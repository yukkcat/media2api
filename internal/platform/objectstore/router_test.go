package objectstore

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/artifact"
	objectstores3 "github.com/yukkcat/media2api/internal/platform/objectstore/s3"
)

func TestRouterLocalCleanupUsesOnlyConfiguredProfiles(t *testing.T) {
	t.Parallel()
	const content = "cloud image"
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Length", fmt.Sprint(len(content)))
		w.Header().Set("ETag", `"test-etag"`)
		w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, content)
		}
	}))
	defer server.Close()
	config := Config{
		LocalRoot: t.TempDir(),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	router, err := NewRouter(ctx, func(context.Context) (Config, error) { return config, nil })
	if err != nil {
		t.Fatal(err)
	}
	if names := router.StoreNames(); !slices.Equal(names, []string{"local"}) {
		t.Fatalf("cleanup stores = %v, want only local", names)
	}
	for _, name := range router.StoreNames() {
		store, err := router.ResolveStore(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.(artifact.ObjectLister).List(ctx, "tenants/", 10); err != nil {
			t.Fatal(err)
		}
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("local cleanup sent %d requests to an unused S3 endpoint", got)
	}
	if _, err := router.ResolveStore(ctx, "s3"); err == nil {
		t.Fatal("accepted an unnamed cloud store")
	}
	config.Profiles = map[string]objectstores3.Config{"images": {
		Endpoint: server.URL, Bucket: "media2api", AccessKey: "test-access", SecretKey: "test-secret",
		Region: "us-east-1", PathStyle: true,
	}}
	store, err := router.SelectStore(ctx, "profile:images", artifact.StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	reader, err := store.Open(ctx, "tenants/t/jobs/j/outputs/image.png")
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(reader)
	_ = reader.Close()
	if err != nil || string(got) != content || requests.Load() == 0 {
		t.Fatalf("configured S3 read = %q, requests = %d, err = %v", got, requests.Load(), err)
	}
}

func TestRouterCleanupCatalogRefreshesConfiguredStores(t *testing.T) {
	config := Config{LocalRoot: t.TempDir()}
	router, err := NewRouter(context.Background(), func(context.Context) (Config, error) { return config, nil })
	if err != nil {
		t.Fatal(err)
	}
	config.Profiles = map[string]objectstores3.Config{"r2": {}, "cos": {}}
	if _, err := router.ResolveStore(context.Background(), "local"); err != nil {
		t.Fatal(err)
	}
	if got, want := router.StoreNames(), []string{"local", "profile:cos", "profile:r2"}; !slices.Equal(got, want) {
		t.Fatalf("enabled cleanup stores = %v, want %v", got, want)
	}
	config.Profiles = nil
	if _, err := router.ResolveStore(context.Background(), "local"); err != nil {
		t.Fatal(err)
	}
	if got := router.StoreNames(); !slices.Equal(got, []string{"local"}) {
		t.Fatalf("disabled cleanup stores = %v, want only local", got)
	}
}
