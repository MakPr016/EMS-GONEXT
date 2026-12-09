package media

import (
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"strings"
	"testing"

	"gonext/internal/config"
	"gonext/internal/secure"
)

// Integration tests against the dev S3 stand-in. Skipped unless GONEXT_IT_S3_ENDPOINT and its
// keys are set (the backup identity, which may create buckets). GONEXT_IT_MEDIA_ACCESS_KEY /
// _SECRET_KEY (the dev media identity) additionally check bucket scoping.
func itStore(t *testing.T, access, secret, bucket string) *S3Store {
	t.Helper()
	ep := os.Getenv("GONEXT_IT_S3_ENDPOINT")
	if ep == "" || access == "" {
		t.Skip("GONEXT_IT_S3_* not set")
	}
	u, _ := url.Parse(ep)
	st, err := NewS3Store(&config.Media{S3Endpoint: u, S3Bucket: bucket, S3AccessKey: access, S3SecretKey: secret})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestIT_S3StoreRoundTrip(t *testing.T) {
	bucket := "it-media-" + strings.ToLower(secure.RandomCrockford(8))
	st := itStore(t, os.Getenv("GONEXT_IT_S3_ACCESS_KEY"), os.Getenv("GONEXT_IT_S3_SECRET_KEY"), bucket)
	ctx := context.Background()
	if err := st.EnsureBucket(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureBucket(ctx); err != nil {
		t.Fatalf("second EnsureBucket: %v", err)
	}
	key := Key(NewID(), "lg")
	data := []byte("\xff\xd8not-really-a-jpeg")
	if err := st.Put(ctx, key, data, "image/jpeg"); err != nil {
		t.Fatal(err)
	}
	o, err := st.Get(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(o.Body)
	_ = o.Body.Close()
	if string(got) != string(data) || o.Size != int64(len(data)) {
		t.Fatalf("round trip: %q (%d)", got, o.Size)
	}
	if err := st.Delete(ctx, key); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Get(ctx, key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
	// Wrong secret: the signature is rejected.
	bad := itStore(t, os.Getenv("GONEXT_IT_S3_ACCESS_KEY"), "wrong-secret", bucket)
	if err := bad.Put(ctx, key, data, "image/jpeg"); err == nil {
		t.Fatal("put with a wrong secret succeeded")
	}
}

func TestIT_S3MediaCredentialsAreScoped(t *testing.T) {
	access, secret := os.Getenv("GONEXT_IT_MEDIA_ACCESS_KEY"), os.Getenv("GONEXT_IT_MEDIA_SECRET_KEY")
	if access == "" {
		t.Skip("GONEXT_IT_MEDIA_ACCESS_KEY not set")
	}
	ctx := context.Background()
	media := itStore(t, access, secret, "gonext-media")
	if err := media.EnsureBucket(ctx); err != nil {
		t.Fatal(err)
	}
	key := Key(NewID(), "md")
	if err := media.Put(ctx, key, []byte("x"), "image/jpeg"); err != nil {
		t.Fatalf("media identity cannot write its own bucket: %v", err)
	}
	_ = media.Delete(ctx, key)
	// Seed a real object with the backup identity (SeaweedFS answers 404 for a missing key before
	// checking permissions), then confirm the media identity gets 403 on every operation.
	admin := itStore(t, os.Getenv("GONEXT_IT_S3_ACCESS_KEY"), os.Getenv("GONEXT_IT_S3_SECRET_KEY"), "gonext-backups")
	if err := admin.EnsureBucket(ctx); err != nil {
		t.Fatal(err)
	}
	probe := "it-scope/" + NewID()
	if err := admin.Put(ctx, probe, []byte("backup-bytes"), "application/octet-stream"); err != nil {
		t.Fatal(err)
	}
	defer admin.Delete(ctx, probe)
	backups := itStore(t, access, secret, "gonext-backups")
	if _, err := backups.Get(ctx, probe); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("media identity read the backup bucket (err=%v)", err)
	}
	if err := backups.Put(ctx, probe+"-evil", []byte("x"), "text/plain"); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("media identity wrote the backup bucket (err=%v)", err)
	}
	if err := backups.Delete(ctx, probe); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("media identity deleted from the backup bucket (err=%v)", err)
	}
}
