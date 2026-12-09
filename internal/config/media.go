package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
)

// Media is the configuration for uploaded images (Phase 2). Images live in their own
// S3-compatible bucket, separate from backups: the app's media credentials must not be able to
// read or write the backup bucket, and the backup credentials never reach app servers.
type Media struct {
	S3Endpoint  *url.URL
	S3Bucket    string
	S3AccessKey string
	S3SecretKey string
	S3Region    string
	// PublicBaseURL, when set, is where browsers load images from (a CDN or public bucket
	// endpoint): "<PublicBaseURL>/<key>". When empty, images are served by GET /api/media/<key>.
	PublicBaseURL string
}

var (
	mediaOnce sync.Once
	media     *Media
	mediaErr  error
)

// LoadMedia returns the validated media configuration. Validated on first use, so routes that
// never touch images keep working while it is unset.
func LoadMedia() (*Media, error) {
	mediaOnce.Do(func() { media, mediaErr = parseMedia(os.Getenv) })
	return media, mediaErr
}

func parseMedia(get Getenv) (*Media, error) {
	var errs []error
	req := func(k string) string {
		v := strings.TrimSpace(get(k))
		if v == "" {
			errs = append(errs, fmt.Errorf("%s is required", k))
		}
		return v
	}
	m := &Media{
		S3Bucket:      req("MEDIA_S3_BUCKET"),
		S3AccessKey:   req("MEDIA_S3_ACCESS_KEY"),
		S3SecretKey:   req("MEDIA_S3_SECRET_KEY"),
		S3Region:      strings.TrimSpace(get("MEDIA_S3_REGION")),
		PublicBaseURL: strings.TrimRight(strings.TrimSpace(get("MEDIA_PUBLIC_BASE_URL")), "/"),
	}
	prod := strings.TrimSpace(get("APP_ENV")) == "production"
	if raw := req("MEDIA_S3_ENDPOINT"); raw != "" {
		u, err := url.Parse(raw)
		switch {
		case err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https"):
			errs = append(errs, errors.New("MEDIA_S3_ENDPOINT must be a URL like https://s3.example.com"))
		case prod && u.Scheme != "https":
			errs = append(errs, errors.New("MEDIA_S3_ENDPOINT must be https in production"))
		default:
			m.S3Endpoint = u
		}
	}
	if m.PublicBaseURL != "" {
		u, err := url.Parse(m.PublicBaseURL)
		if err != nil || u.Host == "" || (u.Scheme != "https" && !(u.Scheme == "http" && !prod)) {
			errs = append(errs, errors.New("MEDIA_PUBLIC_BASE_URL must be an https URL"))
		}
	}
	if b := strings.TrimSpace(get("BACKUP_S3_BUCKET")); b != "" && b == m.S3Bucket {
		errs = append(errs, errors.New("MEDIA_S3_BUCKET must not be the backup bucket"))
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("invalid media configuration: %w", errors.Join(errs...))
	}
	return m, nil
}
