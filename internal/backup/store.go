// Package backup implements encrypted, verified, off-site logical backups (plan Part C):
//
//	mongodump --oplog --archive --gzip  →  age (public recipient)  →  S3 multipart upload
//
// with a JSON manifest per backup, retention pruning, deep verification and restores through a
// scratch mongod (Database Tools refuse --oplogReplay together with namespace renames, see
// docs/backups.md).
package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"gonext/internal/opsenv"
)

// Store is the S3-compatible bucket holding backups.
type Store struct {
	c      *minio.Client
	bucket string
	prefix string
}

// StoreFromEnv builds a Store from BACKUP_S3_* variables.
func StoreFromEnv() (*Store, error) {
	env, err := opsenv.Require("BACKUP_S3_ENDPOINT", "BACKUP_S3_BUCKET", "BACKUP_S3_ACCESS_KEY", "BACKUP_S3_SECRET_KEY")
	if err != nil {
		return nil, err
	}
	return NewStore(env["BACKUP_S3_ENDPOINT"], env["BACKUP_S3_BUCKET"], env["BACKUP_S3_ACCESS_KEY"], env["BACKUP_S3_SECRET_KEY"],
		opsenv.Get("BACKUP_S3_PREFIX", "backups/"))
}

// NewStore connects to an S3 endpoint given as a URL (http:// for local stand-ins).
func NewStore(endpoint, bucket, access, secret, prefix string) (*Store, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("BACKUP_S3_ENDPOINT must be a URL like https://s3.example.com")
	}
	c, err := minio.New(u.Host, &minio.Options{
		Creds:        credentials.NewStaticV4(access, secret, ""),
		Secure:       u.Scheme == "https",
		BucketLookup: minio.BucketLookupPath,
	})
	if err != nil {
		return nil, err
	}
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	return &Store{c: c, bucket: bucket, prefix: prefix}, nil
}

// EnsureBucket creates the bucket if missing (dev/test convenience; production buckets are
// provisioned with their own access policy).
func (s *Store) EnsureBucket(ctx context.Context) error {
	ok, err := s.c.BucketExists(ctx, s.bucket)
	if err != nil {
		return err
	}
	if ok {
		return nil
	}
	return s.c.MakeBucket(ctx, s.bucket, minio.MakeBucketOptions{})
}

func (s *Store) archiveKey(id string) string  { return s.prefix + id + ".archive.gz.age" }
func (s *Store) manifestKey(id string) string { return s.prefix + id + ".manifest.json" }

func (s *Store) putManifest(ctx context.Context, m *Manifest) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	_, err = s.c.PutObject(ctx, s.bucket, s.manifestKey(m.BackupID), strings.NewReader(string(b)), int64(len(b)),
		minio.PutObjectOptions{ContentType: "application/json"})
	return err
}

// Manifest loads one manifest.
func (s *Store) Manifest(ctx context.Context, id string) (*Manifest, error) {
	obj, err := s.c.GetObject(ctx, s.bucket, s.manifestKey(id), minio.GetObjectOptions{})
	if err != nil {
		return nil, err
	}
	defer obj.Close()
	var m Manifest
	if err := json.NewDecoder(obj).Decode(&m); err != nil {
		var er minio.ErrorResponse
		if errors.As(err, &er) && er.Code == "NoSuchKey" {
			return nil, fmt.Errorf("backup %s not found", id)
		}
		return nil, fmt.Errorf("read manifest %s: %w", id, err)
	}
	return &m, nil
}

// List returns every manifest, newest first.
func (s *Store) List(ctx context.Context) ([]Manifest, error) {
	var out []Manifest
	for obj := range s.c.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{Prefix: s.prefix, Recursive: true}) {
		if obj.Err != nil {
			return nil, obj.Err
		}
		if !strings.HasSuffix(obj.Key, ".manifest.json") {
			continue
		}
		id := strings.TrimSuffix(strings.TrimPrefix(obj.Key, s.prefix), ".manifest.json")
		m, err := s.Manifest(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

// openArchive streams the encrypted archive.
func (s *Store) openArchive(ctx context.Context, id string) (io.ReadCloser, error) {
	return s.c.GetObject(ctx, s.bucket, s.archiveKey(id), minio.GetObjectOptions{})
}

// Delete removes a backup's archive and manifest.
func (s *Store) Delete(ctx context.Context, id string) error {
	if err := s.c.RemoveObject(ctx, s.bucket, s.archiveKey(id), minio.RemoveObjectOptions{}); err != nil {
		return err
	}
	return s.c.RemoveObject(ctx, s.bucket, s.manifestKey(id), minio.RemoveObjectOptions{})
}

// putArchiveForTest overwrites an archive object (tamper tests).
func (s *Store) putArchiveForTest(ctx context.Context, id string, data []byte) error {
	_, err := s.c.PutObject(ctx, s.bucket, s.archiveKey(id), strings.NewReader(string(data)), int64(len(data)), minio.PutObjectOptions{})
	return err
}

// Manifest describes one backup.
type Manifest struct {
	BackupID      string            `json:"backupId"`
	CreatedAt     time.Time         `json:"createdAt"`
	Reason        string            `json:"reason"`
	DBName        string            `json:"dbName"`
	SchemaVersion int               `json:"schemaVersion"`
	GitSha        string            `json:"gitSha,omitempty"`
	ToolVersions  map[string]string `json:"toolVersions"`
	Counts        map[string]int64  `json:"counts"` // approximate, taken just before the dump
	SizeBytes     int64             `json:"sizeBytes"`
	SHA256        string            `json:"sha256"` // of the encrypted object
	Encryption    string            `json:"encryption"`
	Oplog         bool              `json:"oplog"`
	Verified      bool              `json:"verified"`
	VerifiedAt    *time.Time        `json:"verifiedAt,omitempty"`
}
