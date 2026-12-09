// Package media stores and serves uploaded images (event covers).
//
// Uploads are decoded, validated and re-encoded server-side (see process.go) so stored files
// never carry the uploader's original bytes or metadata. Objects are immutable: every upload gets
// a new random ID, and replaced covers stay stored because revisions and deleted events still
// refer to them.
package media

import (
	"bytes"
	"context"
	"errors"
	"io"
	"regexp"
	"sync"

	"gonext/internal/config"
)

// ErrNotFound is returned by Store.Get for a missing object.
var ErrNotFound = errors.New("media object not found")

// Object is a stored object being read.
type Object struct {
	Body        io.ReadCloser
	Size        int64
	ContentType string
	ETag        string
}

// Store is the object storage behind media.
type Store interface {
	Put(ctx context.Context, key string, data []byte, contentType string) error
	Get(ctx context.Context, key string) (*Object, error)
	Delete(ctx context.Context, key string) error
}

// KeyPattern matches every key this package writes: covers/<id>/<variant>.jpg.
var KeyPattern = regexp.MustCompile(`^covers/[0-9a-z]{26}/(lg|md|og)\.jpg$`)

// ---------------------------------------------------------------------------------------------
// Memory (tests)
// ---------------------------------------------------------------------------------------------

// MemoryStore keeps objects in memory (tests).
type MemoryStore struct {
	mu   sync.Mutex
	objs map[string][]byte
	// FailPut makes Put fail (tests of the pending → discarded path).
	FailPut bool
}

// NewMemoryStore returns an empty store.
func NewMemoryStore() *MemoryStore { return &MemoryStore{objs: map[string][]byte{}} }

func (m *MemoryStore) Put(_ context.Context, key string, data []byte, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.FailPut {
		return errors.New("injected put failure")
	}
	m.objs[key] = append([]byte(nil), data...)
	return nil
}

func (m *MemoryStore) Get(_ context.Context, key string) (*Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.objs[key]
	if !ok {
		return nil, ErrNotFound
	}
	return &Object{Body: io.NopCloser(bytes.NewReader(b)), Size: int64(len(b)), ContentType: "image/jpeg"}, nil
}

func (m *MemoryStore) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.objs, key)
	return nil
}

// Has reports whether key exists (tests).
func (m *MemoryStore) Has(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.objs[key]
	return ok
}

// Len is the number of stored objects (tests).
func (m *MemoryStore) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.objs)
}

// ---------------------------------------------------------------------------------------------
// Shared instance
// ---------------------------------------------------------------------------------------------

var (
	sharedMu    sync.Mutex
	sharedStore Store
)

// Shared returns the process-wide store built from configuration.
func Shared() (Store, *config.Media, error) {
	cfg, err := config.LoadMedia()
	if err != nil {
		return nil, nil, err
	}
	sharedMu.Lock()
	defer sharedMu.Unlock()
	if sharedStore == nil {
		s, err := NewS3Store(cfg)
		if err != nil {
			return nil, nil, err
		}
		sharedStore = s
	}
	return sharedStore, cfg, nil
}

// URL is where a browser loads key from.
func URL(cfg *config.Media, key string) string {
	if cfg != nil && cfg.PublicBaseURL != "" {
		return cfg.PublicBaseURL + "/" + key
	}
	return "/api/media/" + key
}
