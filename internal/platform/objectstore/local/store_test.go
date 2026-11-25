package local

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/yukkcat/media2api/internal/artifact"
)

func TestStorePutOpenAndDelete(t *testing.T) {
	t.Parallel()

	store := newTestStore(t)
	content := []byte("durable image bytes")
	stored, err := store.Put(context.Background(), artifact.PutRequest{
		Key:      "tenants/t/jobs/j/outputs/0000-artifact",
		Body:     bytes.NewReader(content),
		MaxBytes: 1024,
	})
	if err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	if stored.SizeBytes != int64(len(content)) || stored.ChecksumSHA256 != sha256.Sum256(content) {
		t.Fatalf("stored Object = %+v", stored)
	}
	reader, err := store.Open(context.Background(), stored.Key)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	got, readErr := io.ReadAll(reader)
	closeErr := reader.Close()
	if readErr != nil || closeErr != nil || !bytes.Equal(got, content) {
		t.Fatalf("opened Object = %q, read error = %v, close error = %v", got, readErr, closeErr)
	}
	if err := store.Delete(context.Background(), stored.Key); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if err := store.Delete(context.Background(), stored.Key); err != nil {
		t.Fatalf("idempotent Delete() error = %v", err)
	}
	if _, err := store.Open(context.Background(), stored.Key); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Open(deleted) error = %v, want not exist", err)
	}
}

func TestStoreConcurrentSameBytesIsIdempotent(t *testing.T) {
	t.Parallel()

	store := newTestStore(t)
	content := bytes.Repeat([]byte("same"), 1024)
	const workers = 32
	start := make(chan struct{})
	errorsFound := make(chan error, workers)
	objects := make(chan artifact.StoredObject, workers)
	var wait sync.WaitGroup
	wait.Add(workers)
	for range workers {
		go func() {
			defer wait.Done()
			<-start
			stored, err := store.Put(context.Background(), artifact.PutRequest{
				Key:      "concurrent/same-object",
				Body:     bytes.NewReader(content),
				MaxBytes: int64(len(content)),
			})
			if err != nil {
				errorsFound <- err
				return
			}
			objects <- stored
		}()
	}
	close(start)
	wait.Wait()
	close(errorsFound)
	close(objects)
	for err := range errorsFound {
		t.Errorf("concurrent Put() error = %v", err)
	}
	wantChecksum := sha256.Sum256(content)
	count := 0
	for stored := range objects {
		count++
		if stored.SizeBytes != int64(len(content)) || stored.ChecksumSHA256 != wantChecksum {
			t.Errorf("concurrent stored Object = %+v", stored)
		}
	}
	if count != workers {
		t.Fatalf("successful concurrent puts = %d, want %d", count, workers)
	}
}

func TestStoreRejectsDifferentBytesAtExistingKey(t *testing.T) {
	t.Parallel()

	store := newTestStore(t)
	key := "conflict/object"
	if _, err := store.Put(context.Background(), artifact.PutRequest{Key: key, Body: bytes.NewReader([]byte("first")), MaxBytes: 10}); err != nil {
		t.Fatalf("first Put() error = %v", err)
	}
	if _, err := store.Put(context.Background(), artifact.PutRequest{Key: key, Body: bytes.NewReader([]byte("second")), MaxBytes: 10}); !errors.Is(err, artifact.ErrObjectConflict) {
		t.Fatalf("conflicting Put() error = %v, want Object conflict", err)
	}
	reader, err := store.Open(context.Background(), key)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	content, _ := io.ReadAll(reader)
	_ = reader.Close()
	if string(content) != "first" {
		t.Fatalf("conflict replaced immutable Object with %q", content)
	}
}

func TestStoreRejectsOversizeWithoutPublishing(t *testing.T) {
	t.Parallel()

	store := newTestStore(t)
	key := "bounded/object"
	if _, err := store.Put(context.Background(), artifact.PutRequest{
		Key: key, Body: bytes.NewReader([]byte("too large")), MaxBytes: 3,
	}); !errors.Is(err, artifact.ErrObjectTooLarge) {
		t.Fatalf("oversize Put() error = %v, want byte-limit error", err)
	}
	if _, err := store.Open(context.Background(), key); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Open(oversize) error = %v, want not exist", err)
	}
}

func TestStorePublishesVerifiedStagingObjectIdempotently(t *testing.T) {
	t.Parallel()

	store := newTestStore(t)
	content := []byte("verified image bytes")
	staged, err := store.Put(context.Background(), artifact.PutRequest{
		Key: "staging/session", Body: bytes.NewReader(content), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatalf("Put(staging) error = %v", err)
	}
	published, err := store.Publish(context.Background(), staged, "tenants/t/inputs/art/content")
	if err != nil {
		t.Fatalf("Publish() error = %v", err)
	}
	if published.Key != "tenants/t/inputs/art/content" || published.SizeBytes != staged.SizeBytes || published.ChecksumSHA256 != staged.ChecksumSHA256 {
		t.Fatalf("published Object = %+v", published)
	}
	if err := store.Delete(context.Background(), staged.Key); err != nil {
		t.Fatalf("Delete(staging) error = %v", err)
	}
	if replayed, err := store.Publish(context.Background(), staged, published.Key); err != nil || replayed != published {
		t.Fatalf("idempotent Publish() = %+v, %v", replayed, err)
	}
	reader, err := store.Open(context.Background(), published.Key)
	if err != nil {
		t.Fatalf("Open(published) error = %v", err)
	}
	got, _ := io.ReadAll(reader)
	_ = reader.Close()
	if !bytes.Equal(got, content) {
		t.Fatalf("published bytes = %q", got)
	}
}

func TestStorePublishRejectsConflictingDestination(t *testing.T) {
	t.Parallel()

	store := newTestStore(t)
	staged, err := store.Put(context.Background(), artifact.PutRequest{
		Key: "staging/session", Body: bytes.NewReader([]byte("first")), MaxBytes: 10,
	})
	if err != nil {
		t.Fatalf("Put(staging) error = %v", err)
	}
	if _, err := store.Put(context.Background(), artifact.PutRequest{
		Key: "inputs/art/content", Body: bytes.NewReader([]byte("other")), MaxBytes: 10,
	}); err != nil {
		t.Fatalf("Put(destination) error = %v", err)
	}
	if _, err := store.Publish(context.Background(), staged, "inputs/art/content"); !errors.Is(err, artifact.ErrObjectConflict) {
		t.Fatalf("Publish(conflict) error = %v, want Object conflict", err)
	}
}

func TestStorePublishHandlesStagingCleanupAfterPathResolution(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"matching destination", "conflicting destination", "missing destination"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			store := newTestStore(t)
			content := []byte("verified image bytes")
			staged, err := store.Put(context.Background(), artifact.PutRequest{
				Key: "staging/session", Body: bytes.NewReader(content), MaxBytes: 1024,
			})
			if err != nil {
				t.Fatal(err)
			}
			const destinationKey = "inputs/art/content"
			source, sourceErr := store.resolveExisting(staged.Key)
			destination, parent, err := store.resolveForWrite(destinationKey)
			if sourceErr != nil || err != nil {
				t.Fatalf("resolve publication paths: %v, %v", sourceErr, err)
			}
			expected := artifact.StoredObject{Key: destinationKey, SizeBytes: staged.SizeBytes, ChecksumSHA256: staged.ChecksumSHA256}
			// Another publisher finishes and removes the staging key while this
			// caller retains its successfully resolved source path.
			switch state {
			case "matching destination":
				if _, err := store.Publish(context.Background(), staged, destinationKey); err != nil {
					t.Fatal(err)
				}
			case "conflicting destination":
				if _, err := store.Put(context.Background(), artifact.PutRequest{Key: destinationKey, Body: bytes.NewReader(bytes.Repeat([]byte("x"), len(content))), MaxBytes: 1024}); err != nil {
					t.Fatal(err)
				}
			}
			if err := store.Delete(context.Background(), staged.Key); err != nil {
				t.Fatal(err)
			}
			result, err := store.publishResolved(staged, expected, source, destination, parent, sourceErr)
			switch state {
			case "matching destination":
				if err != nil || result != expected {
					t.Fatalf("publication after staging cleanup = %+v, %v; want %+v", result, err, expected)
				}
			case "conflicting destination":
				if !errors.Is(err, artifact.ErrObjectConflict) {
					t.Fatalf("publication after staging cleanup = %+v, %v; want Object conflict", result, err)
				}
			case "missing destination":
				if !errors.Is(err, artifact.ErrObjectNotFound) {
					t.Fatalf("publication after staging cleanup = %+v, %v; want Object not found", result, err)
				}
			}
		})
	}
}

func TestStoreRejectsUnsafeKeys(t *testing.T) {
	t.Parallel()

	store := newTestStore(t)
	keys := []string{"", "/absolute", "../escape", "a/../escape", "a\\escape", "C:/escape", "a//b", "./a"}
	for _, key := range keys {
		key := key
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			_, err := store.Put(context.Background(), artifact.PutRequest{Key: key, Body: bytes.NewReader([]byte("x")), MaxBytes: 1})
			if err == nil {
				t.Fatalf("Put(%q) unexpectedly succeeded", key)
			}
		})
	}
}

func TestStoreHonorsCanceledContext(t *testing.T) {
	t.Parallel()

	store := newTestStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := store.Put(ctx, artifact.PutRequest{Key: "canceled/object", Body: bytes.NewReader([]byte("x")), MaxBytes: 1})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Put(canceled) error = %v, want context cancellation", err)
	}
}

func newTestStore(t *testing.T) *Store {
	t.Helper()
	root := filepath.Join(t.TempDir(), "objects")
	store, err := New(root)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return store
}
