package media

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"gonext/internal/config"
)

// S3Store stores objects in an S3-compatible bucket using path-style requests signed with AWS
// Signature Version 4.
//
// It is deliberately a small standard-library client rather than minio-go: this package is
// compiled into the Next.js Go route executable, and minio-go pulls in
// golang.org/x/net/publicsuffix, whose go:embed data files the Next Go builder cannot resolve
// from the module cache. The ops CLIs (internal/backup) still use minio-go.
type S3Store struct {
	endpoint *url.URL
	bucket   string
	access   string
	secret   string
	region   string
	client   *http.Client
	now      func() time.Time
}

// NewS3Store builds a client for the bucket described by cfg.
func NewS3Store(cfg *config.Media) (*S3Store, error) {
	if cfg.S3Endpoint == nil {
		return nil, fmt.Errorf("media: S3 endpoint missing")
	}
	region := cfg.S3Region
	if region == "" {
		region = "us-east-1"
	}
	return &S3Store{
		endpoint: cfg.S3Endpoint, bucket: cfg.S3Bucket, access: cfg.S3AccessKey, secret: cfg.S3SecretKey, region: region,
		client: &http.Client{Timeout: 60 * time.Second}, now: time.Now,
	}, nil
}

var emptySHA = hex.EncodeToString(sha256.New().Sum(nil))

// objectURL is <endpoint>/<bucket>/<key> (path style). Keys are validated by KeyPattern, but
// each segment is escaped anyway.
func (s *S3Store) objectURL(key string) *url.URL {
	segs := []string{s.bucket}
	if key != "" {
		segs = append(segs, strings.Split(key, "/")...)
	}
	esc := make([]string, len(segs))
	for i, seg := range segs {
		esc[i] = awsEscape(seg)
	}
	base := strings.TrimRight(s.endpoint.Path, "/")
	u := *s.endpoint
	u.Path = base + "/" + strings.Join(segs, "/")
	u.RawPath = base + "/" + strings.Join(esc, "/")
	u.RawQuery = ""
	return &u
}

// awsEscape percent-encodes everything except unreserved characters (RFC 3986), as SigV4
// requires for canonical URIs.
func awsEscape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func hmacSHA256(key []byte, msg string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(msg))
	return m.Sum(nil)
}

// sign adds SigV4 headers to req. payloadHash is the hex SHA-256 of the body.
func (s *S3Store) sign(req *http.Request, payloadHash string) {
	t := s.now().UTC()
	amzDate := t.Format("20060102T150405Z")
	day := t.Format("20060102")
	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("x-amz-content-sha256", payloadHash)
	req.Header.Set("Host", req.URL.Host)

	names := []string{"host"}
	for k := range req.Header {
		lk := strings.ToLower(k)
		if lk != "host" && (strings.HasPrefix(lk, "x-amz-") || lk == "content-type" || lk == "cache-control") {
			names = append(names, lk)
		}
	}
	sort.Strings(names)
	var canonHeaders strings.Builder
	for _, n := range names {
		v := req.URL.Host
		if n != "host" {
			v = strings.TrimSpace(req.Header.Get(n))
		}
		canonHeaders.WriteString(n + ":" + v + "\n")
	}
	signed := strings.Join(names, ";")
	canonReq := strings.Join([]string{req.Method, req.URL.EscapedPath(), req.URL.RawQuery, canonHeaders.String(), signed, payloadHash}, "\n")
	scope := day + "/" + s.region + "/s3/aws4_request"
	sum := sha256.Sum256([]byte(canonReq))
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(sum[:])
	k := hmacSHA256([]byte("AWS4"+s.secret), day)
	k = hmacSHA256(k, s.region)
	k = hmacSHA256(k, "s3")
	k = hmacSHA256(k, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(k, toSign))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+s.access+"/"+scope+", SignedHeaders="+signed+", Signature="+sig)
}

func (s *S3Store) do(ctx context.Context, method, key string, body []byte, hdr map[string]string) (*http.Response, error) {
	var rd io.Reader
	hash := emptySHA
	if body != nil {
		rd = bytes.NewReader(body)
		sum := sha256.Sum256(body)
		hash = hex.EncodeToString(sum[:])
	}
	req, err := http.NewRequestWithContext(ctx, method, s.objectURL(key).String(), rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.ContentLength = int64(len(body))
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	s.sign(req, hash)
	return s.client.Do(req)
}

func s3Error(op string, res *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(res.Body, 2048))
	_ = res.Body.Close()
	msg := string(b)
	if i := strings.Index(msg, "<Code>"); i >= 0 {
		if j := strings.Index(msg[i:], "</Code>"); j > 0 {
			msg = msg[i+6 : i+j]
		}
	}
	return fmt.Errorf("s3 %s: HTTP %d %s", op, res.StatusCode, strings.TrimSpace(msg))
}

func (s *S3Store) Put(ctx context.Context, key string, data []byte, contentType string) error {
	res, err := s.do(ctx, http.MethodPut, key, data, map[string]string{
		"Content-Type": contentType, "Cache-Control": "public, max-age=31536000, immutable",
	})
	if err != nil {
		return err
	}
	if res.StatusCode/100 != 2 {
		return s3Error("put", res)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	return res.Body.Close()
}

func (s *S3Store) Get(ctx context.Context, key string) (*Object, error) {
	res, err := s.do(ctx, http.MethodGet, key, nil, nil)
	if err != nil {
		return nil, err
	}
	switch {
	case res.StatusCode == http.StatusNotFound:
		_ = res.Body.Close()
		return nil, ErrNotFound
	case res.StatusCode/100 != 2:
		return nil, s3Error("get", res)
	}
	return &Object{Body: res.Body, Size: res.ContentLength, ContentType: res.Header.Get("Content-Type"), ETag: res.Header.Get("ETag")}, nil
}

func (s *S3Store) Delete(ctx context.Context, key string) error {
	res, err := s.do(ctx, http.MethodDelete, key, nil, nil)
	if err != nil {
		return err
	}
	if res.StatusCode/100 != 2 && res.StatusCode != http.StatusNotFound {
		return s3Error("delete", res)
	}
	return res.Body.Close()
}

// EnsureBucket creates the bucket if missing (dev/test convenience; production buckets are
// provisioned with their own policy).
func (s *S3Store) EnsureBucket(ctx context.Context) error {
	res, err := s.do(ctx, http.MethodHead, "", nil, nil)
	if err != nil {
		return err
	}
	_ = res.Body.Close()
	if res.StatusCode/100 == 2 {
		return nil
	}
	if res.StatusCode != http.StatusNotFound {
		return fmt.Errorf("s3 head bucket: HTTP %d", res.StatusCode)
	}
	var body []byte
	if s.region != "us-east-1" {
		body = []byte(`<CreateBucketConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><LocationConstraint>` +
			s.region + `</LocationConstraint></CreateBucketConfiguration>`)
	}
	res, err = s.do(ctx, http.MethodPut, "", body, nil)
	if err != nil {
		return err
	}
	if res.StatusCode/100 != 2 {
		return s3Error("create bucket", res)
	}
	return res.Body.Close()
}
