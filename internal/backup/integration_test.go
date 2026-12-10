package backup

// End-to-end backup/restore against the dev stack. Skipped unless GONEXT_IT_MONGO_URI (root) and
// GONEXT_IT_S3_ENDPOINT are set, e.g.
//   GONEXT_IT_MONGO_URI="mongodb://root:rootdev@localhost:27027/?authSource=admin&directConnection=true"
//   GONEXT_IT_S3_ENDPOINT=http://localhost:9100 GONEXT_IT_S3_ACCESS_KEY=backupdev GONEXT_IT_S3_SECRET_KEY=backupdev-secret

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"go.mongodb.org/mongo-driver/v2/bson"

	"gonext/internal/db"
	"gonext/internal/maintenance"
	"gonext/internal/secure"
)

func TestIT_BackupRestoreRoundTrip(t *testing.T) {
	mongoURI := os.Getenv("GONEXT_IT_MONGO_URI")
	endpoint := os.Getenv("GONEXT_IT_S3_ENDPOINT")
	if mongoURI == "" || endpoint == "" {
		t.Skip("GONEXT_IT_MONGO_URI / GONEXT_IT_S3_ENDPOINT not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	store, err := NewStore(endpoint, "gonext-it", os.Getenv("GONEXT_IT_S3_ACCESS_KEY"), os.Getenv("GONEXT_IT_S3_SECRET_KEY"),
		"it-"+strings.ToLower(secure.RandomCrockford(6))+"/")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.EnsureBucket(ctx); err != nil {
		t.Fatal(err)
	}

	// Seed a source database.
	client, err := db.Connect(mongoURI, 4)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Disconnect(ctx)
	src := "itbk_" + strings.ToLower(secure.RandomCrockford(6))
	sdb := client.Database(src)
	defer sdb.Drop(context.Background())
	docs := make([]any, 300)
	for i := range docs {
		docs[i] = bson.M{"i": i}
	}
	if _, err := sdb.Collection("orders").InsertMany(ctx, docs); err != nil {
		t.Fatal(err)
	}
	if _, err := sdb.Collection("events").InsertOne(ctx, bson.M{"title": "x"}); err != nil {
		t.Fatal(err)
	}

	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	idFile := filepath.Join(t.TempDir(), "key.txt")
	if err := os.WriteFile(idFile, []byte(id.String()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cr := &Creator{Store: store, MongoURI: mongoURI, DBName: src, Recipient: id.Recipient().String()}
	m, err := cr.Create(ctx, "integration test")
	if err != nil {
		t.Fatal(err)
	}
	if !m.Verified || m.Counts["orders"] != 300 || m.SizeBytes == 0 {
		t.Fatalf("unexpected manifest %+v", m)
	}

	rs := &Restorer{Store: store, TargetURI: mongoURI, IdentityFile: idFile}
	if err := rs.VerifyDeep(ctx, m.BackupID); err != nil {
		t.Fatalf("deep verify: %v", err)
	}

	target := src + "_r"
	tdb := client.Database(target)
	defer tdb.Drop(context.Background())
	rep, err := rs.Restore(ctx, m.BackupID, RestoreOptions{TargetDB: target})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Mismatches) != 0 || rep.Counts["orders"] != 300 || rep.Counts["events"] != 1 {
		t.Fatalf("restore report %+v", rep)
	}
	st, err := maintenance.Read(ctx, tdb)
	if err != nil || !st.Enabled || st.By != "restore" {
		t.Fatalf("maintenance must be on in the restored target: %+v %v", st, err)
	}

	// Non-empty target without overwrite flags is refused.
	if _, err := rs.Restore(ctx, m.BackupID, RestoreOptions{TargetDB: target}); !errors.Is(err, ErrTargetNotEmpty) {
		t.Fatalf("expected ErrTargetNotEmpty, got %v", err)
	}

	// Wrong identity fails cleanly at decryption.
	other, _ := age.GenerateX25519Identity()
	otherFile := filepath.Join(t.TempDir(), "other.txt")
	_ = os.WriteFile(otherFile, []byte(other.String()+"\n"), 0o600)
	bad := &Restorer{Store: store, TargetURI: mongoURI, IdentityFile: otherFile}
	if err := bad.VerifyDeep(ctx, m.BackupID); err == nil || !strings.Contains(err.Error(), "decrypt") {
		t.Fatalf("wrong identity: expected decrypt error, got %v", err)
	}

	// Tampered archive (one byte flipped) fails the SHA-256 check before decryption.
	obj, _ := store.openArchive(ctx, m.BackupID)
	buf := new(strings.Builder)
	_, _ = ioCopy(buf, obj)
	obj.Close()
	data := []byte(buf.String())
	data[len(data)/2] ^= 0xff
	if err := store.putArchiveForTest(ctx, m.BackupID, data); err != nil {
		t.Fatal(err)
	}
	if err := rs.VerifyDeep(ctx, m.BackupID); err == nil || !strings.Contains(err.Error(), "integrity check failed") {
		t.Fatalf("tampered archive: expected integrity failure, got %v", err)
	}
	_ = store.Delete(ctx, m.BackupID)
}
