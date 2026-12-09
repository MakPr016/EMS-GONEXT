package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/minio/minio-go/v7"
	"github.com/oklog/ulid/v2"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"gonext/internal/db"
	"gonext/internal/schema"
)

// Creator takes backups.
type Creator struct {
	Store     *Store
	Tools     Tools
	MongoURI  string // backup user; cluster-scope `backup` role (required by --oplog)
	DBName    string
	Recipient string // age public key (age1…)
	Now       func() time.Time
	Log       io.Writer
}

func (c *Creator) logf(format string, a ...any) {
	if c.Log != nil {
		fmt.Fprintf(c.Log, format+"\n", a...)
	}
}

// countingHasher writes to w while hashing and counting the bytes that were written.
type countingHasher struct {
	w io.Writer
	h io.Writer
	n int64
}

func (c *countingHasher) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.h.Write(p[:n])
	c.n += int64(n)
	return n, err
}

// Create dumps the whole deployment with --oplog, encrypts, uploads, verifies and records it.
func (c *Creator) Create(ctx context.Context, reason string) (*Manifest, error) {
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	recipient, err := age.ParseX25519Recipient(c.Recipient)
	if err != nil {
		return nil, fmt.Errorf("BACKUP_AGE_RECIPIENT: %w", err)
	}
	versions, err := c.Tools.Versions(ctx)
	if err != nil {
		return nil, err
	}
	client, err := db.Connect(c.MongoURI, 4)
	if err != nil {
		return nil, err
	}
	defer client.Disconnect(context.WithoutCancel(ctx))
	appDB := client.Database(c.DBName)

	m := &Manifest{
		BackupID:     ulid.Make().String(),
		CreatedAt:    now().UTC(),
		Reason:       reason,
		DBName:       c.DBName,
		ToolVersions: versions,
		Encryption:   "age",
		Oplog:        true,
		GitSha:       gitSha(),
	}
	if m.Counts, err = approxCounts(ctx, appDB); err != nil {
		return nil, fmt.Errorf("collect counts: %w", err)
	}
	if m.SchemaVersion, err = schema.AppliedVersion(ctx, appDB); err != nil {
		return nil, fmt.Errorf("read schema version: %w", err)
	}
	c.logf("backup %s: dumping (schema v%d)", m.BackupID, m.SchemaVersion)

	// mongodump → age → (hash, count) → pipe → S3
	pr, pw := io.Pipe()
	hasher := sha256.New()
	ch := &countingHasher{w: pw, h: hasher}
	dumpErr := make(chan error, 1)
	go func() {
		err := func() error {
			enc, err := age.Encrypt(ch, recipient)
			if err != nil {
				return err
			}
			if err := c.Tools.runWithIO(ctx, nil, enc, "mongodump", c.MongoURI, "--oplog", "--archive", "--gzip"); err != nil {
				return err
			}
			return enc.Close()
		}()
		pw.CloseWithError(err)
		dumpErr <- err
	}()
	_, upErr := c.Store.c.PutObject(ctx, c.Store.bucket, c.Store.archiveKey(m.BackupID), pr, -1,
		minio.PutObjectOptions{ContentType: "application/octet-stream", PartSize: 16 << 20})
	_ = pr.CloseWithError(upErr)
	derr := <-dumpErr
	if derr != nil || upErr != nil {
		_ = c.Store.Delete(context.WithoutCancel(ctx), m.BackupID)
		return nil, fmt.Errorf("backup %s failed: %w", m.BackupID, errors.Join(derr, upErr))
	}
	m.SizeBytes = ch.n
	m.SHA256 = hex.EncodeToString(hasher.Sum(nil))
	if err := c.Store.putManifest(ctx, m); err != nil {
		return nil, err
	}
	c.logf("backup %s: uploaded %d bytes, verifying", m.BackupID, m.SizeBytes)

	if err := c.Store.VerifyStored(ctx, m); err != nil {
		return m, fmt.Errorf("backup %s uploaded but verification failed: %w", m.BackupID, err)
	}
	t := now().UTC()
	m.Verified, m.VerifiedAt = true, &t
	if err := c.Store.putManifest(ctx, m); err != nil {
		return m, err
	}
	if _, err := appDB.Collection(db.CollBackups).InsertOne(ctx, bson.M{
		"backupId": m.BackupID, "createdAt": m.CreatedAt, "reason": m.Reason, "verified": true,
		"sizeBytes": m.SizeBytes, "sha256": m.SHA256, "schemaVersion": m.SchemaVersion,
	}); err != nil {
		c.logf("warning: could not record backups row: %v", err)
	}
	c.logf("backup %s: verified", m.BackupID)
	return m, nil
}

// VerifyStored re-downloads the encrypted object and checks its size and SHA-256 against the
// manifest.
func (s *Store) VerifyStored(ctx context.Context, m *Manifest) error {
	obj, err := s.openArchive(ctx, m.BackupID)
	if err != nil {
		return err
	}
	defer obj.Close()
	h := sha256.New()
	n, err := io.Copy(h, obj)
	if err != nil {
		return err
	}
	if n != m.SizeBytes {
		return fmt.Errorf("size mismatch: stored %d, manifest %d", n, m.SizeBytes)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != m.SHA256 {
		return fmt.Errorf("sha256 mismatch: stored %s, manifest %s", got, m.SHA256)
	}
	return nil
}

func approxCounts(ctx context.Context, d *mongo.Database) (map[string]int64, error) {
	names, err := d.ListCollectionNames(ctx, bson.M{"type": "collection"})
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for _, n := range names {
		if strings.HasPrefix(n, "system.") {
			continue
		}
		cnt, err := d.Collection(n).EstimatedDocumentCount(ctx)
		if err != nil {
			return nil, err
		}
		out[n] = cnt
	}
	return out, nil
}

func gitSha() string {
	out, err := exec.Command("git", "rev-parse", "--short", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
