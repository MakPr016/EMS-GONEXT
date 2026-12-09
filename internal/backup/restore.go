package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"

	"filippo.io/age"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"gonext/internal/db"
	"gonext/internal/maintenance"
	"gonext/internal/secure"
)

// ErrTargetNotEmpty is returned when restoring into a database that already has collections.
var ErrTargetNotEmpty = errors.New("target database exists and is not empty; pass --into-existing --i-understand-this-overwrites to overwrite")

// Restorer restores backups into a new database.
type Restorer struct {
	Store        *Store
	Tools        Tools
	TargetURI    string // restorer user on the restore target deployment
	IdentityFile string // age private key (BACKUP_AGE_IDENTITY_FILE)
	ScratchURI   string // a disposable mongod for --oplogReplay; empty = start one with Docker
	ScratchImage string // default mongo:8.0
	Log          io.Writer
}

// RestoreOptions selects what to restore and where.
type RestoreOptions struct {
	TargetDB     string
	IntoExisting bool     // requires the explicit overwrite acknowledgement at the CLI
	Collections  []string // partial/forensic restore
}

// RestoreReport summarises a restore.
type RestoreReport struct {
	BackupID   string
	TargetDB   string
	Counts     map[string]int64
	Expected   map[string]int64
	Mismatches []string
	Duration   time.Duration
}

func (r *Restorer) logf(format string, a ...any) {
	if r.Log != nil {
		fmt.Fprintf(r.Log, format+"\n", a...)
	}
}

// DefaultTargetName is <db>_restore_<yyyymmddhhmm>.
func DefaultTargetName(dbName string, now time.Time) string {
	return fmt.Sprintf("%s_restore_%s", dbName, now.UTC().Format("200601021504"))
}

// Restore downloads and checks the archive (SHA-256 before any decryption), replays it with
// --oplogReplay into a scratch mongod, copies the application database into the target under
// its new name, and turns maintenance on in the target.
func (r *Restorer) Restore(ctx context.Context, id string, o RestoreOptions) (*RestoreReport, error) {
	start := time.Now()
	m, err := r.Store.Manifest(ctx, id)
	if err != nil {
		return nil, err
	}
	if !m.Verified {
		return nil, fmt.Errorf("backup %s is not verified", id)
	}
	if o.TargetDB == "" {
		return nil, errors.New("target database name required")
	}

	target, err := db.Connect(r.TargetURI, 4)
	if err != nil {
		return nil, err
	}
	defer target.Disconnect(context.WithoutCancel(ctx))
	tdb := target.Database(o.TargetDB)
	existing, err := tdb.ListCollectionNames(ctx, bson.M{})
	if err != nil {
		return nil, fmt.Errorf("inspect target: %w", err)
	}
	if len(existing) > 0 && !o.IntoExisting {
		return nil, ErrTargetNotEmpty
	}

	// 1. Download to a temp file and verify before decrypting anything.
	tmp, err := os.CreateTemp("", "gonext-restore-*.age")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if err := r.downloadVerified(ctx, m, tmp); err != nil {
		return nil, err
	}
	r.logf("archive verified (sha256 %s…)", m.SHA256[:12])

	ids, err := r.identities()
	if err != nil {
		return nil, err
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	plain, err := age.Decrypt(tmp, ids...)
	if err != nil {
		return nil, fmt.Errorf("decrypt: %w", err)
	}

	// 2. Replay the whole-deployment dump into a scratch mongod.
	scratchURI, stopScratch, err := r.scratch(ctx)
	if err != nil {
		return nil, err
	}
	defer stopScratch()
	r.logf("replaying into scratch mongod")
	if err := r.Tools.runWithIO(ctx, plain, nil, "mongorestore", scratchURI, "--archive", "--gzip", "--oplogReplay"); err != nil {
		return nil, err
	}

	// 3. Copy the app database from scratch into the target under its new name.
	r.logf("copying %s → %s", m.DBName, o.TargetDB)
	pr, pw := io.Pipe()
	dumpErr := make(chan error, 1)
	go func() {
		err := r.Tools.runWithIO(ctx, nil, pw, "mongodump", scratchURI, "--db="+m.DBName, "--archive")
		pw.CloseWithError(err)
		dumpErr <- err
	}()
	args := []string{"--archive", "--nsFrom=" + m.DBName + ".*", "--nsTo=" + o.TargetDB + ".*"}
	for _, c := range o.Collections {
		args = append(args, "--nsInclude="+m.DBName+"."+c)
	}
	if o.IntoExisting {
		args = append(args, "--drop")
	}
	restoreErr := r.Tools.runWithIO(ctx, pr, nil, "mongorestore", r.TargetURI, args...)
	_ = pr.CloseWithError(restoreErr)
	if err := errors.Join(<-dumpErr, restoreErr); err != nil {
		return nil, err
	}

	// 4. Maintenance on in the target immediately, before any verification (plan R4 §1.1a).
	if err := maintenance.Write(ctx, tdb, maintenance.State{
		Enabled: true, Message: "Restoring", Since: time.Now().UTC(), By: "restore",
	}); err != nil {
		return nil, fmt.Errorf("set maintenance in target: %w", err)
	}

	rep := &RestoreReport{BackupID: id, TargetDB: o.TargetDB, Expected: m.Counts}
	if rep.Counts, err = exactCounts(ctx, tdb); err != nil {
		return nil, err
	}
	for coll, want := range m.Counts {
		if len(o.Collections) > 0 && !contains(o.Collections, coll) {
			continue
		}
		if got := rep.Counts[coll]; got != want {
			rep.Mismatches = append(rep.Mismatches, fmt.Sprintf("%s: manifest≈%d restored=%d", coll, want, got))
		}
	}
	rep.Duration = time.Since(start)
	return rep, nil
}

func (r *Restorer) downloadVerified(ctx context.Context, m *Manifest, dst io.Writer) error {
	obj, err := r.Store.openArchive(ctx, m.BackupID)
	if err != nil {
		return err
	}
	defer obj.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, h), obj)
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	if n != m.SizeBytes || hex.EncodeToString(h.Sum(nil)) != m.SHA256 {
		return fmt.Errorf("archive integrity check failed (size %d/%d, sha256 mismatch=%v); refusing to decrypt",
			n, m.SizeBytes, hex.EncodeToString(h.Sum(nil)) != m.SHA256)
	}
	return nil
}

func (r *Restorer) identities() ([]age.Identity, error) {
	if r.IdentityFile == "" {
		return nil, errors.New("BACKUP_AGE_IDENTITY_FILE is required for restore")
	}
	f, err := os.Open(r.IdentityFile)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return age.ParseIdentities(f)
}

// scratch returns a URI for a disposable mongod, starting a Docker container if none was given.
func (r *Restorer) scratch(ctx context.Context) (string, func(), error) {
	if r.ScratchURI != "" {
		return r.ScratchURI, func() {}, nil
	}
	image := r.ScratchImage
	if image == "" {
		image = "mongo:8.0"
	}
	port, err := freePort()
	if err != nil {
		return "", nil, err
	}
	name := "gonext-scratch-" + strings.ToLower(secure.RandomCrockford(8))
	out, err := exec.CommandContext(ctx, "docker", "run", "-d", "--rm", "--name", name,
		"-p", fmt.Sprintf("127.0.0.1:%d:27017", port), image).CombinedOutput()
	if err != nil {
		return "", nil, fmt.Errorf("start scratch mongod (docker): %w: %s", err, strings.TrimSpace(string(out)))
	}
	stop := func() { _ = exec.Command("docker", "stop", name).Run() }
	uri := fmt.Sprintf("mongodb://127.0.0.1:%d/?directConnection=true", port)
	c, err := db.Connect(uri, 1)
	if err != nil {
		stop()
		return "", nil, err
	}
	defer c.Disconnect(context.WithoutCancel(ctx))
	deadline := time.Now().Add(60 * time.Second)
	for {
		pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err = c.Ping(pctx, nil)
		cancel()
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			stop()
			return "", nil, fmt.Errorf("scratch mongod did not start: %w", err)
		}
		time.Sleep(500 * time.Millisecond)
	}
	return uri, stop, nil
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

func exactCounts(ctx context.Context, d *mongo.Database) (map[string]int64, error) {
	names, err := d.ListCollectionNames(ctx, bson.M{"type": "collection"})
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for _, n := range names {
		if strings.HasPrefix(n, "system.") {
			continue
		}
		c, err := d.Collection(n).CountDocuments(ctx, bson.M{})
		if err != nil {
			return nil, err
		}
		out[n] = c
	}
	return out, nil
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// VerifyDeep downloads, checks, decrypts and dry-runs a restore of the archive.
func (r *Restorer) VerifyDeep(ctx context.Context, id string) error {
	m, err := r.Store.Manifest(ctx, id)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp("", "gonext-verify-*.age")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if err := r.downloadVerified(ctx, m, tmp); err != nil {
		return err
	}
	ids, err := r.identities()
	if err != nil {
		return err
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	plain, err := age.Decrypt(tmp, ids...)
	if err != nil {
		return fmt.Errorf("decrypt: %w", err)
	}
	return r.Tools.runWithIO(ctx, plain, nil, "mongorestore", r.TargetURI, "--archive", "--gzip", "--dryRun")
}
