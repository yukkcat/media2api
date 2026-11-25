package postgres

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/clock"
	"github.com/yukkcat/media2api/internal/media"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/testkit"
)

type providerInputQueryStub struct {
	row    postgresdb.ResolveProviderInputArtifactRow
	err    error
	called postgresdb.ResolveProviderInputArtifactParams
}

func (stub *providerInputQueryStub) ResolveProviderInputArtifact(_ context.Context, params postgresdb.ResolveProviderInputArtifactParams) (postgresdb.ResolveProviderInputArtifactRow, error) {
	stub.called = params
	return stub.row, stub.err
}

type resolverObjectStore struct {
	objects map[string][]byte
}

func (store *resolverObjectStore) Put(_ context.Context, request artifact.PutRequest) (artifact.StoredObject, error) {
	data, err := io.ReadAll(io.LimitReader(request.Body, request.MaxBytes+1))
	if err != nil {
		return artifact.StoredObject{}, err
	}
	if int64(len(data)) > request.MaxBytes {
		return artifact.StoredObject{}, artifact.ErrObjectTooLarge
	}
	checksum := sha256.Sum256(data)
	if store.objects == nil {
		store.objects = make(map[string][]byte)
	}
	store.objects[request.Key] = append([]byte(nil), data...)
	return artifact.StoredObject{Key: request.Key, SizeBytes: int64(len(data)), ChecksumSHA256: checksum}, nil
}

func (store *resolverObjectStore) Open(_ context.Context, key string) (io.ReadCloser, error) {
	data, ok := store.objects[key]
	if !ok {
		return nil, artifact.ErrObjectNotFound
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (store *resolverObjectStore) Delete(_ context.Context, key string) error {
	delete(store.objects, key)
	return nil
}

func TestInputArtifactResolverAuthorizesBoundInputAndReturnsBoundedIntegrityReader(t *testing.T) {
	t.Parallel()
	content := []byte("input-content")
	checksum := sha256.Sum256(content)
	mediaType := "image/png"
	size := int64(len(content))
	query := &providerInputQueryStub{row: postgresdb.ResolveProviderInputArtifactRow{
		ID: "01ARZ3NDEKTSV4RRFFQ69G5FB0", TenantID: resolverSnapshot("OPENAI").TenantID,
		Kind: "INPUT", ContentStatus: string(artifact.ContentAvailable), RetentionStatus: "RETAINED",
		Store: "local", ObjectKey: "tenants/tenant/inputs/art/content", MediaType: &mediaType,
		SizeBytes: &size, ChecksumSha256: checksum[:],
	}}
	store := &resolverObjectStore{objects: map[string][]byte{"tenants/tenant/inputs/art/content": content}}
	resolver, err := newInputArtifactResolver(query, InputArtifactResolverConfig{StoreName: "local", Store: store, MaxBytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := resolverSnapshot("OPENAI")
	input, err := resolver.Open(context.Background(), snapshot, media.ArtifactReference{ArtifactID: "art_01ARZ3NDEKTSV4RRFFQ69G5FB0"})
	if err != nil {
		t.Fatalf("Open() error = %v query=%+v objects=%v", err, query.called, store.objects)
	}
	if query.called.TenantID != snapshot.TenantID || query.called.JobID != snapshot.JobID || query.called.ArtifactID != "01ARZ3NDEKTSV4RRFFQ69G5FB0" {
		t.Fatalf("query params = %+v", query.called)
	}
	if input.MediaType != mediaType || input.SizeBytes != size || input.Reader == nil {
		t.Fatalf("Input = %+v", input)
	}
	got, readErr := io.ReadAll(input.Reader)
	closeErr := input.Reader.Close()
	if readErr != nil || closeErr != nil || !bytes.Equal(got, content) {
		t.Fatalf("read input = %q, readErr=%v closeErr=%v", got, readErr, closeErr)
	}
}

func TestInputArtifactResolverFailsClosedForBindingStateAndStorePolicy(t *testing.T) {
	t.Parallel()
	snapshot := resolverSnapshot("OPENAI")
	content := []byte("content")
	checksum := sha256.Sum256(content)
	mediaType := "image/png"
	size := int64(len(content))
	base := postgresdb.ResolveProviderInputArtifactRow{
		ID: "01ARZ3NDEKTSV4RRFFQ69G5FB0", TenantID: snapshot.TenantID,
		Kind: "INPUT", ContentStatus: string(artifact.ContentAvailable), RetentionStatus: "RETAINED",
		Store: "local", ObjectKey: "inputs/art/content", MediaType: &mediaType,
		SizeBytes: &size, ChecksumSha256: checksum[:],
	}
	for _, test := range []struct {
		name string
		row  postgresdb.ResolveProviderInputArtifactRow
		err  error
		max  int64
	}{
		{name: "not found", row: base, err: pgx.ErrNoRows, max: 1024},
		{name: "wrong tenant", row: func() postgresdb.ResolveProviderInputArtifactRow {
			value := base
			value.TenantID = "01ARZ3NDEKTSV4RRFFQ69G5FBA"
			return value
		}(), max: 1024},
		{name: "wrong kind", row: func() postgresdb.ResolveProviderInputArtifactRow { value := base; value.Kind = "OUTPUT"; return value }(), max: 1024},
		{name: "transferring", row: func() postgresdb.ResolveProviderInputArtifactRow {
			value := base
			value.ContentStatus = string(artifact.ContentTransferring)
			return value
		}(), max: 1024},
		{name: "deleted retention", row: func() postgresdb.ResolveProviderInputArtifactRow {
			value := base
			value.RetentionStatus = "DELETED"
			return value
		}(), max: 1024},
		{name: "wrong store", row: func() postgresdb.ResolveProviderInputArtifactRow { value := base; value.Store = "r2"; return value }(), max: 1024},
		{name: "oversized", row: base, max: 2},
		{name: "missing media type", row: func() postgresdb.ResolveProviderInputArtifactRow { value := base; value.MediaType = nil; return value }(), max: 1024},
		{name: "bad checksum", row: func() postgresdb.ResolveProviderInputArtifactRow {
			value := base
			value.ChecksumSha256 = []byte("short")
			return value
		}(), max: 1024},
		{name: "expired", row: func() postgresdb.ResolveProviderInputArtifactRow {
			value := base
			value.ExpiresAt = pgtype.Timestamptz{Time: time.Now().Add(-time.Minute), Valid: true}
			return value
		}(), max: 1024},
	} {
		test := test
		t.Run(test.name, func(t *testing.T) {
			query := &providerInputQueryStub{row: test.row, err: test.err}
			resolver, resolverErr := newInputArtifactResolver(query, InputArtifactResolverConfig{StoreName: "local", Store: &resolverObjectStore{objects: map[string][]byte{base.ObjectKey: content}}, MaxBytes: test.max})
			if resolverErr != nil {
				t.Fatal(resolverErr)
			}
			_, openErr := resolver.Open(context.Background(), snapshot, media.ArtifactReference{ArtifactID: "art_01ARZ3NDEKTSV4RRFFQ69G5FB0"})
			if !errors.Is(openErr, ErrInputArtifactUnavailable) {
				t.Fatalf("Open() error = %v, want opaque unavailable", openErr)
			}
		})
	}
}

func TestInputArtifactResolverDetectsTruncatedChangedAndGrownObjects(t *testing.T) {
	t.Parallel()
	snapshot := resolverSnapshot("OPENAI")
	content := []byte("input-content")
	checksum := sha256.Sum256(content)
	mediaType := "image/png"
	size := int64(len(content))
	row := postgresdb.ResolveProviderInputArtifactRow{
		ID: "01ARZ3NDEKTSV4RRFFQ69G5FB0", TenantID: snapshot.TenantID,
		Kind: "INPUT", ContentStatus: string(artifact.ContentAvailable), RetentionStatus: "RETAINED",
		Store: "local", ObjectKey: "inputs/art/content", MediaType: &mediaType,
		SizeBytes: &size, ChecksumSha256: checksum[:],
	}
	for _, data := range [][]byte{content[:len(content)-1], append(append([]byte(nil), content...), '!'), bytes.Replace(content, []byte("content"), []byte("tampered"), 1)} {
		query := &providerInputQueryStub{row: row}
		store := &resolverObjectStore{objects: map[string][]byte{row.ObjectKey: data}}
		resolver, err := newInputArtifactResolver(query, InputArtifactResolverConfig{StoreName: "local", Store: store, MaxBytes: 1024})
		if err != nil {
			t.Fatal(err)
		}
		input, err := resolver.Open(context.Background(), snapshot, media.ArtifactReference{ArtifactID: "art_01ARZ3NDEKTSV4RRFFQ69G5FB0"})
		if err != nil {
			t.Fatal(err)
		}
		_, readErr := io.ReadAll(input.Reader)
		_ = input.Reader.Close()
		if !errors.Is(readErr, ErrInputArtifactIntegrity) {
			t.Fatalf("data %q read error = %v, want integrity error", data, readErr)
		}
	}
}

func TestInputArtifactResolverHonorsCanceledContext(t *testing.T) {
	t.Parallel()
	query := &providerInputQueryStub{}
	resolver, err := newInputArtifactResolver(query, InputArtifactResolverConfig{StoreName: "local", Store: &resolverObjectStore{}, MaxBytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = resolver.Open(ctx, resolverSnapshot("OPENAI"), media.ArtifactReference{ArtifactID: "art_01ARZ3NDEKTSV4RRFFQ69G5FB0"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Open() error = %v, want context.Canceled", err)
	}
}

func TestInputArtifactResolverUsesConfiguredClockForExpiry(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	manual := testkit.NewManualClock(now)
	content := []byte("input-content")
	checksum := sha256.Sum256(content)
	mediaType := "image/png"
	size := int64(len(content))
	expires := now.Add(time.Minute)
	row := postgresdb.ResolveProviderInputArtifactRow{
		ID: "01ARZ3NDEKTSV4RRFFQ69G5FB0", TenantID: resolverSnapshot("OPENAI").TenantID,
		Kind: "INPUT", ContentStatus: string(artifact.ContentAvailable), RetentionStatus: "RETAINED",
		Store: "local", ObjectKey: "inputs/art/content", MediaType: &mediaType,
		SizeBytes: &size, ChecksumSha256: checksum[:], ExpiresAt: pgtype.Timestamptz{Time: expires, Valid: true},
	}
	query := &providerInputQueryStub{row: row}
	store := &resolverObjectStore{objects: map[string][]byte{row.ObjectKey: content}}
	resolver, err := newInputArtifactResolver(query, InputArtifactResolverConfig{
		StoreName: "local", Store: store, MaxBytes: 1024, Clock: manual,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := resolver.Open(context.Background(), resolverSnapshot("OPENAI"), media.ArtifactReference{ArtifactID: "art_01ARZ3NDEKTSV4RRFFQ69G5FB0"}); err != nil {
		t.Fatalf("Open() before expiry: %v", err)
	}
	manual.Advance(2 * time.Minute)
	if _, err := resolver.Open(context.Background(), resolverSnapshot("OPENAI"), media.ArtifactReference{ArtifactID: "art_01ARZ3NDEKTSV4RRFFQ69G5FB0"}); !errors.Is(err, ErrInputArtifactUnavailable) {
		t.Fatalf("Open() after configured expiry = %v, want unavailable", err)
	}
	var _ clock.Clock = manual
}

func TestInputFilenameAddsMIMEExtensionWithoutChangingSafeNames(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		objectKey string
		mediaType string
		want      string
	}{
		{name: "content key gets png", objectKey: "inputs/art/content", mediaType: "image/png", want: "content.png"},
		{name: "content key gets jpeg", objectKey: "inputs/art/content", mediaType: "image/jpeg; charset=binary", want: "content.jpg"},
		{name: "existing matching extension remains", objectKey: "inputs/art/source.webp", mediaType: "image/webp", want: "source.webp"},
		{name: "existing extension follows MIME", objectKey: "inputs/art/source.bin", mediaType: "image/gif", want: "source.gif"},
		{name: "unknown MIME keeps extension", objectKey: "inputs/art/source.bin", mediaType: "image/x-custom", want: "source.bin"},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			if got := inputFilename(test.objectKey, test.mediaType); got != test.want {
				t.Fatalf("inputFilename(%q, %q) = %q, want %q", test.objectKey, test.mediaType, got, test.want)
			}
		})
	}
}

var _ provider.InputResolver = (*InputArtifactResolver)(nil)
