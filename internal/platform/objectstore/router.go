package objectstore

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yukkcat/media2api/internal/artifact"
	objectstorelocal "github.com/yukkcat/media2api/internal/platform/objectstore/local"
	objectstores3 "github.com/yukkcat/media2api/internal/platform/objectstore/s3"
)

// Router keeps input writes local and resolves output/reader stores by name.
// Config is loaded from persisted settings; clients are reused until it changes.
type Router struct {
	config     func(context.Context) (Config, error)
	mu         sync.Mutex
	hash       [32]byte
	local      artifact.StagingStore
	profiles   map[string]artifact.StagingStore
	profileErr map[string]error
}

func NewRouter(ctx context.Context, config func(context.Context) (Config, error)) (*Router, error) {
	if config == nil {
		return nil, fmt.Errorf("Object Store configuration resolver is required")
	}
	router := &Router{config: config}
	if _, err := router.backends(ctx); err != nil {
		return nil, err
	}
	return router, nil
}

func (r *Router) backends(ctx context.Context) (artifact.StagingStore, error) {
	config, err := r.config(ctx)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(config)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(raw)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.local != nil && hash == r.hash {
		return r.local, nil
	}
	local, err := objectstorelocal.NewWithConfig(objectstorelocal.Config{
		Root: config.LocalRoot, PublicEndpoint: config.LocalPublicEndpoint, SigningKey: config.LocalSigningKey,
	})
	if err != nil {
		return nil, err
	}
	profiles := make(map[string]artifact.StagingStore)
	profileErrs := make(map[string]error)
	for id, profileConfig := range config.Profiles {
		if strings.TrimSpace(id) == "" || strings.TrimSpace(id) != id || strings.ContainsAny(id, "\x00\r\n") {
			return nil, fmt.Errorf("Object Store profile id is invalid")
		}
		profileStore, profileErr := objectstores3.New(profileConfig)
		profiles[id], profileErrs[id] = profileStore, profileErr
	}
	r.hash, r.local, r.profiles, r.profileErr = hash, local, profiles, profileErrs
	return local, nil
}

func (r *Router) StoreNames() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	names := []string{"local"}
	profileStart := len(names)
	for id := range r.profiles {
		names = append(names, "profile:"+id)
	}
	sort.Strings(names[profileStart:])
	return names
}

func (r *Router) ResolveStore(ctx context.Context, name string) (artifact.StagingStore, error) {
	return r.SelectStore(ctx, name, artifact.StoreOptions{UploadTimeout: 30 * time.Second})
}

func (r *Router) SelectStore(ctx context.Context, name string, options artifact.StoreOptions) (artifact.StagingStore, error) {
	if name != "local" && !strings.HasPrefix(name, "profile:") {
		return nil, fmt.Errorf("unknown Object Store %q", name)
	}
	local, err := r.backends(ctx)
	if err != nil {
		return nil, err
	}
	if name == "local" {
		return local, nil
	}
	id := strings.TrimPrefix(name, "profile:")
	r.mu.Lock()
	store, ok := r.profiles[id]
	profileErr := r.profileErr[id]
	r.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("unknown Object Store profile %q", id)
	}
	if profileErr != nil {
		return nil, fmt.Errorf("Object Store profile %q is unavailable: %w", id, profileErr)
	}
	return &timeoutStore{StagingStore: store, timeout: options.UploadTimeout}, nil
}

func (r *Router) Put(ctx context.Context, request artifact.PutRequest) (artifact.StoredObject, error) {
	store, err := r.ResolveStore(ctx, "local")
	if err != nil {
		return artifact.StoredObject{}, err
	}
	return store.Put(ctx, request)
}

func (r *Router) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	store, err := r.ResolveStore(ctx, "local")
	if err != nil {
		return nil, err
	}
	return store.Open(ctx, key)
}

func (r *Router) Delete(ctx context.Context, key string) error {
	store, err := r.ResolveStore(ctx, "local")
	if err != nil {
		return err
	}
	return store.Delete(ctx, key)
}

func (r *Router) Publish(ctx context.Context, staged artifact.StoredObject, destination string) (artifact.StoredObject, error) {
	store, err := r.ResolveStore(ctx, "local")
	if err != nil {
		return artifact.StoredObject{}, err
	}
	return store.Publish(ctx, staged, destination)
}

func (r *Router) PresignGet(ctx context.Context, key string, ttl time.Duration) (artifact.SignedURL, error) {
	store, err := r.ResolveStore(ctx, "local")
	if err != nil {
		return artifact.SignedURL{}, err
	}
	if signer, ok := store.(artifact.URLSigner); ok {
		return signer.PresignGet(ctx, key, ttl)
	}
	return artifact.SignedURL{}, artifact.ErrURLSigningUnavailable
}

// Only local stores issue URLs served by this process. Endpoint changes do not
// change the signing key or the private root used to verify existing URLs.
func (r *Router) VerifySignedURL(key string, expires int64, signature string) bool {
	r.mu.Lock()
	local := r.local
	r.mu.Unlock()
	verifier, ok := local.(interface {
		VerifySignedURL(string, int64, string) bool
	})
	return ok && verifier.VerifySignedURL(key, expires, signature)
}

type timeoutStore struct {
	artifact.StagingStore
	timeout time.Duration
}

func uploadContext(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, timeout)
}
func (s *timeoutStore) Put(ctx context.Context, request artifact.PutRequest) (artifact.StoredObject, error) {
	ctx, cancel := uploadContext(ctx, s.timeout)
	defer cancel()
	return s.StagingStore.Put(ctx, request)
}
func (s *timeoutStore) Publish(ctx context.Context, staged artifact.StoredObject, destination string) (artifact.StoredObject, error) {
	ctx, cancel := uploadContext(ctx, s.timeout)
	defer cancel()
	return s.StagingStore.Publish(ctx, staged, destination)
}
func (s *timeoutStore) PresignGet(ctx context.Context, key string, ttl time.Duration) (artifact.SignedURL, error) {
	if signer, ok := s.StagingStore.(artifact.URLSigner); ok {
		return signer.PresignGet(ctx, key, ttl)
	}
	return artifact.SignedURL{}, artifact.ErrURLSigningUnavailable
}

var _ artifact.StoreCatalog = (*Router)(nil)
var _ artifact.StoreSelector = (*Router)(nil)
var _ artifact.StagingStore = (*Router)(nil)
